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

// keyedKinds are the letters of the rows that are elements of a list the body holds and that a write names by their own
// id. The other elements are positional rows, named by their position in their list.
const keyedKinds = "FRP"

// becameRow is a row as a contract_row write left it: the seq of the write, the research or reproduce step it names, and
// the value it stored.
type becameRow struct {
	seq         int64
	step, value string
}

// becameLists are the positional rows of a contract as its row writes left them, by the letter of their list. Entry p of a
// list is the row at position p, or nil for a position no write stored a row at.
type becameLists map[byte][]*becameRow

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
// belongs to the step its newest contract_row write names, and is listed only while the body its contract holds now still
// holds it as that write left it; see listedRows. The contracts are the design's contracts, in position order, and then its
// drafts, and the rows of each contract are in the order they were written. A design no record holds has none.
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
	record, err := s.cfg.Store.Contract(ctx, contract)
	if err != nil && !errors.Is(err, store.ErrNoContract) {
		return nil, fmt.Errorf("read contract %s: %w", contract, err)
	}
	body, err := s.currentBody(ctx, contract, record)
	if err != nil {
		return nil, err
	}
	versions := make(map[int64]string, len(record.Versions))
	for _, version := range record.Versions {
		versions[version.Version] = version.Body
	}
	return listedRows(writes, body, versions)
}

// currentBody returns the body contract holds now: its draft, else its working copy, else its newest version of record. A
// contract that holds none of them has an empty body.
func (s *Service) currentBody(
	ctx context.Context,
	contract string,
	record store.ContractRecord,
) (store.ContractBody, error) {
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
	newest, ok := newestVersion(record.Versions)
	if !ok {
		return store.ContractBody{}, nil
	}
	return store.ContractBody{Body: newest.Body, Decisions: newest.Decisions}, nil
}

// listedRows returns the rows of one contract that its writes name a research or reproduce step for and that current still
// holds with the value the write stored, oldest first by seq. versions holds the body of each version of the contract, by
// its number. A keyed row is held where current holds its id with its value. A positional row is held where the lists
// rebased onto current hold it, so a row current holds at another position or with another value is not listed, and
// neither is a row whose newest write names no step.
func listedRows(
	writes []store.ContractRowWrite,
	current store.ContractBody,
	versions map[int64]string,
) ([]listedRow, error) {
	ops := rowOps(writes)
	held, err := heldRows(current)
	if err != nil {
		return nil, err
	}
	var listed []listedRow
	for id, row := range replayKeyed(ops) {
		now, ok := held[id]
		if row.step == "" || !ok || !sameValue(row.value, now.value) {
			continue
		}
		listed = append(listed, listedRow{seq: row.seq, step: row.step, row: id, text: now.text})
	}
	lists, err := replayLists(ops, versions)
	if err != nil {
		return nil, err
	}
	rows, err := positionalRows(current.Body)
	if err != nil {
		return nil, err
	}
	for kind, body := range rows {
		for index, row := range rebaseRows(lists[kind], body) {
			if row == nil || row.step == "" {
				continue
			}
			listed = append(listed, listedRow{
				seq: row.seq, step: row.step, row: rowID(kind, index), text: body[index].text,
			})
		}
	}
	slices.SortFunc(listed, func(a, b listedRow) int { return cmp.Compare(a.seq, b.seq) })
	return listed, nil
}

// rowOps returns the writes that change a contract's rows, oldest first, as its body applied them: a strike is replaced by
// the removals it made, as strikeRows gives them, and a keep is left out, since a keep changes no row.
func rowOps(writes []store.ContractRowWrite) []store.ContractRowWrite {
	var ops []store.ContractRowWrite
	for len(writes) > 0 {
		switch writes[0].Action {
		case store.RowActionStrike:
			rows, used := strikeRows(writes)
			for _, row := range rows {
				ops = append(ops, store.ContractRowWrite{
					Seq: writes[0].Seq, Version: writes[0].Version, Row: row, Action: store.RowActionRemove,
				})
			}
			writes = writes[used:]
		case store.RowActionWrite, store.RowActionRemove:
			ops = append(ops, writes[0])
			writes = writes[1:]
		default:
			writes = writes[1:]
		}
	}
	return ops
}

// strikeRows returns the rows the strike at the head of writes removes, in the order the body removes them, and how many
// writes the strike takes. The strike removes its addition and each row a remove write names it in depends for: the store
// writes those removals right after the strike, over the same version. The body removes the highest numbered row of a list
// first, so each removal's number still names the row it removed, and the replay does the same.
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

// versionGroups splits ops into runs of consecutive ops made over the same version, oldest first. A draft's writes are made
// over version 0, and each working copy's writes over the version it was copied from.
func versionGroups(ops []store.ContractRowWrite) [][]store.ContractRowWrite {
	var groups [][]store.ContractRowWrite
	for _, op := range ops {
		last := len(groups) - 1
		if last >= 0 && groups[last][0].Version == op.Version {
			groups[last] = append(groups[last], op)
			continue
		}
		groups = append(groups, []store.ContractRowWrite{op})
	}
	return groups
}

// replayKeyed returns the rows ops leave that a write names by their own id: the F, R, P and D rows and each section. A
// removal takes its row out, and a later write of an id names its row.
func replayKeyed(ops []store.ContractRowWrite) map[string]becameRow {
	keyed := make(map[string]becameRow)
	for _, op := range ops {
		if _, _, positional := positionalRow(op.Row); positional {
			continue
		}
		if op.Action == store.RowActionRemove {
			delete(keyed, op.Row)
			continue
		}
		keyed[op.Row] = becameRow{seq: op.Seq, step: op.Step, value: op.Value}
	}
	return keyed
}

// replayLists replays the positional writes of ops and returns the lists they leave. A version's writes apply to that
// version's body, so each version's body the replay reaches is the base its lists are rebased onto before its writes.
// A draft's writes apply to the draft as it was before its first write, which no record holds, so they are replayed with
// padding: see applyRows.
func replayLists(ops []store.ContractRowWrite, versions map[int64]string) (becameLists, error) {
	lists := make(becameLists)
	for _, group := range versionGroups(ops) {
		version := group[0].Version
		if version == 0 {
			applyRows(lists, group, true)
			continue
		}
		if body, known := versions[version]; known {
			bases, err := positionalRows(body)
			if err != nil {
				return nil, err
			}
			for kind, rows := range bases {
				lists[kind] = rebaseRows(lists[kind], rows)
			}
		}
		applyRows(lists, group, false)
	}
	return lists, nil
}

// applyRows applies the positional writes of group to lists, each to the list its row is in. A write past the end of its
// list appends its row, as the body does, and a removal takes its row out and moves the later rows down one place. When pad
// is set, a list is first padded with rows no write stored, up to the position the write names: the body held those rows
// before the group's first write, and a write names the position its row has in the body.
func applyRows(lists becameLists, group []store.ContractRowWrite, pad bool) {
	for _, op := range group {
		kind, index, positional := positionalRow(op.Row)
		if !positional {
			continue
		}
		list := lists[kind]
		if pad {
			need := index
			if op.Action == store.RowActionRemove {
				need = index + 1
			}
			list = padRows(list, need)
		}
		lists[kind] = applyPositionalRow(list, index, op)
	}
}

// padRows returns list padded with nil rows up to n entries.
func padRows(list []*becameRow, n int) []*becameRow {
	for len(list) < n {
		list = append(list, nil)
	}
	return list
}

// applyPositionalRow returns list with the write op applied to the row at index: a write sets the row there, or appends it
// when index is past the end, and a removal takes the row out, moving the later rows down one place. A removal past the end
// leaves list as it is.
func applyPositionalRow(list []*becameRow, index int, op store.ContractRowWrite) []*becameRow {
	if op.Action == store.RowActionRemove {
		if index < len(list) {
			return slices.Delete(list, index, index+1)
		}
		return list
	}
	row := &becameRow{seq: op.Seq, step: op.Step, value: op.Value}
	if index < len(list) {
		list[index] = row
		return list
	}
	return append(list, row)
}

// rebaseRows returns the rows a list holds as a body holds the positional rows rows: position p keeps the row a write left
// there when the body holds the value that write stored at p, and holds none otherwise.
func rebaseRows(list []*becameRow, rows []heldRow) []*becameRow {
	kept := make([]*becameRow, len(rows))
	for index, row := range rows {
		if index < len(list) && list[index] != nil && sameValue(list[index].value, row.value) {
			kept[index] = list[index]
		}
	}
	return kept
}

// positionalRow returns the letter of the list a positional row is in and its index in that list, counted from 0, and false
// for any other row.
func positionalRow(row string) (byte, int, bool) {
	kind, number, numbered := parseRow(row)
	if !numbered || strings.IndexByte(positionalKinds, kind) < 0 {
		return 0, 0, false
	}
	return kind, number - 1, true
}

// positionalRows returns the rows of each A, N, L and S list body holds, in the order the list holds them, by the list's
// letter.
func positionalRows(body string) (map[byte][]heldRow, error) {
	contract, err := decodeBody(body)
	if err != nil {
		return nil, err
	}
	rows := make(map[byte][]heldRow, len(positionalKinds))
	for index := range len(positionalKinds) {
		kind := positionalKinds[index]
		list, listErr := listRowsOf(contract, kind)
		if listErr != nil {
			return nil, listErr
		}
		rows[kind] = list
	}
	return rows, nil
}

// listRowsOf returns the rows of the list of kind in contract, in the order the list holds them.
func listRowsOf(contract *v1.EpicContract, kind byte) ([]heldRow, error) {
	message := contract.ProtoReflect()
	field := message.Descriptor().Fields().ByJSONName(rowListName(kind))
	list := message.Get(field).List()
	rows := make([]heldRow, 0, list.Len())
	for index := range list.Len() {
		element := list.Get(index)
		value, err := listElementValue(field, element)
		if err != nil {
			return nil, err
		}
		rows = append(rows, heldRow{value: value, text: listElementText(kind, element)})
	}
	return rows, nil
}

// heldRows returns the rows body holds that a write names by their own id: each F, R and P element by its id, each
// decision by its id, and each top-level section of the contract by its JSON name. Each holds the value the body encodes it
// as, which a write stores, and its text.
func heldRows(body store.ContractBody) (map[string]heldRow, error) {
	contract, err := decodeBody(body.Body)
	if err != nil {
		return nil, err
	}
	held := make(map[string]heldRow)
	for index := range len(keyedKinds) {
		err = heldKeyedRows(held, contract, keyedKinds[index])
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

// heldKeyedRows adds each element of the list of kind to held by the element's own id.
func heldKeyedRows(held map[string]heldRow, contract *v1.EpicContract, kind byte) error {
	message := contract.ProtoReflect()
	field := message.Descriptor().Fields().ByJSONName(rowListName(kind))
	list := message.Get(field).List()
	for index := range list.Len() {
		element := list.Get(index)
		value, err := listElementValue(field, element)
		if err != nil {
			return err
		}
		held[messageID(element.Message())] = heldRow{value: value, text: listElementText(kind, element)}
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

// sameValue reports whether the JSON values a and b are the same value, whatever their spacing and key order. A value that
// is not JSON is the same as none.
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
