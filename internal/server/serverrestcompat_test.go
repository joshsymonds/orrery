package server_test

import (
	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"slices"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented contract, design and step the compatibility tests seed. Their rows are stored at compatStart and a
// second after it, at fixed unix seconds, so no test reads the wall clock.
const (
	compatContract = "synthetic-repo/compat"
	compatDesign   = "synthetic-compat-design"
	compatStep     = "step-compat-research"
	compatDoing    = "Read the failure rows"
	compatStart    = int64(1_700_000_800)
)

// compatRowWriteSQL stores a row write with the columns 00107 gave contract_row_writes. A row write stored before 00175
// has no step, value or rated, so the statement names none of them.
const compatRowWriteSQL = `INSERT INTO contract_row_writes (contract, seq, version, row, action, depends, words, maker,
	quote, maker_reason, delegation, session, at) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)`

// compatRawExec runs query with args on the store file at path through a raw handle, closed when it returns. The tests
// use it to store rows the store's own writes do not store, such as rows from before a migration.
func compatRawExec(t *testing.T, path, query string, args ...any) {
	t.Helper()
	raw, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open raw handle: %v", err)
	}
	defer func() {
		if err := raw.Close(); err != nil {
			t.Errorf("close raw handle: %v", err)
		}
	}()
	if _, err := pgtest.ExecContext(t.Context(), raw, query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// compatStoreOlderRowWrite stores, at path, session's write of F1 of compatContract at at, as a row write stored before
// 00175 holds it: version 1, no step, no value and no rating.
func compatStoreOlderRowWrite(t *testing.T, path, session string, at int64) {
	t.Helper()
	compatRawExec(t, path, compatRowWriteSQL, compatContract, 1, 1, "F1", "write", "", "Synthetic failure.", "", "",
		"", "", session, at)
}

// compatStoreWorkingCopy stores, at path, the working copy of compatContract over version 1 with body, as a store from
// before 00175 holds one: written by contractWriterB at contractTimeB, with no decisions.
func compatStoreWorkingCopy(t *testing.T, path string, body *enginev1.EpicContract) {
	t.Helper()
	encoded, err := protojson.Marshal(body)
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	compatRawExec(t, path, `INSERT INTO contract_working (contract, version, body, decisions, writer, created, updated)
		VALUES ($1, 1, $2, '[]', $3, $4, $5)`,
		compatContract, string(encoded), contractWriterB, contractTimeB, contractTimeB)
}

// TestServerRestCompatFailureWithOlderWritesServesNoRated checks that an F row held only by a working copy, whose row
// writes all predate 00175, serves no rated failure: those writes set no rating, and no version holds the row.
func TestServerRestCompatFailureWithOlderWritesServesNoRated(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	// The proposed version holds no failure, so F1 is only in the working copy the older write left.
	proposed := contractTestBody(compatContract, "Synthetic compat", "serious")
	proposed.Failures = nil
	proposal := contractTestVersion(t, proposed, 1, contractWriterA, "Synthetic proposal.", contractTimeA, nil)
	if err := st.ProposeContract(t.Context(), compatContract, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	compatStoreWorkingCopy(t, path, contractTestBody(compatContract, "Synthetic compat", "serious"))
	compatStoreOlderRowWrite(t, path, contractWriterB, contractTimeB)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: compatContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if rated := reply.Msg.GetRated(); len(rated) != 0 {
		t.Fatalf("rated = %v, want none", rated)
	}
	rows := reply.Msg.GetRows()
	if len(rows) != 1 || rows[0].GetRow() != "F1" || rows[0].GetStep() != "" {
		t.Fatalf("rows = %v, want the F1 write with no step", rows)
	}
}

// TestServerRestCompatFailureWithNoRowWriteServesWholeVersion checks that an F row no row write names is rated by the
// version that proposed it, which names its writer, with no seq and no maker.
func TestServerRestCompatFailureWithNoRowWriteServesWholeVersion(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	proposal := contractTestVersion(t, contractTestBody(compatContract, "Synthetic compat", "serious"), 1,
		contractWriterA, "Synthetic proposal.", contractTimeA, nil)
	if err := st.ProposeContract(t.Context(), compatContract, proposal); err != nil {
		t.Fatalf("ProposeContract: %v", err)
	}
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))

	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: compatContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if rows := reply.Msg.GetRows(); len(rows) != 0 {
		t.Fatalf("rows = %v, want none", rows)
	}
	assertProtos(t, "rated", reply.Msg.GetRated(), []*orreryv1.ContractFailureRated{{
		Row: "F1", Version: 1, Writer: contractWriterA, Words: "Synthetic proposal.", Time: contractTimeA,
	}})
}

// TestServerRestCompatDesignStepStoredBeforeReadsNoBecameNoDoing checks that a running design step stored before 00175
// reads with no became and no doing, though the contract it reads holds a row that an older write, naming no step, set.
func TestServerRestCompatDesignStepStoredBeforeReadsNoBecameNoDoing(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	seedStepEndsDesign(t, st, compatDesign)
	seedStepEndsStep(t, st, compatDesign, stepEndsStep{id: compatStep, kind: store.StepResearch})
	proposal := contractTestVersion(t, contractTestBody(compatContract, "Synthetic compat", "serious"), 1,
		designSession, "Propose the contract.", compatStart, nil)
	if err := st.ProposeContractInDesign(t.Context(), compatDesign, compatContract, proposal); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
	compatStoreOlderRowWrite(t, path, designSession, compatStart+1)

	got := stepEndsStepOf(t, st, path, compatDesign)
	if got.GetStatus() != "running" || len(got.GetBecame()) != 0 || got.GetDoing() != "" {
		t.Fatalf("step = %v, want running with no became and no doing", got)
	}
}

// compatSeedNewFields seeds the invented design compatDesign in st: its research step runs with the doing line
// compatDoing, and its contract, proposed into it with F1 rated serious, has F1 rated severe through that step by the
// design's conversation. The write sets the rating, names the step and carries a maker.
func compatSeedNewFields(t *testing.T, st *store.Store) {
	t.Helper()
	seedStepEndsDesign(t, st, compatDesign)
	seedStepEndsStep(t, st, compatDesign, stepEndsStep{id: compatStep, kind: store.StepResearch})
	setDoing(t, st, compatStep, compatDoing)
	proposal := contractTestVersion(t, contractTestBody(compatContract, "Synthetic compat", "serious"), 1,
		designSession, "Propose the contract.", compatStart, nil)
	if err := st.ProposeContractInDesign(t.Context(), compatDesign, compatContract, proposal); err != nil {
		t.Fatalf("ProposeContractInDesign: %v", err)
	}
	severe := contractTestBody(compatContract, "Synthetic compat", "serious")
	severe.Failures[0].Rating = "severe"
	encoded, err := protojson.Marshal(severe)
	if err != nil {
		t.Fatalf("Marshal body: %v", err)
	}
	value := becameServeValue(t, severe.GetFailures()[0])
	if _, _, err = st.WriteContractRow(t.Context(), store.ContractRowChange{
		Contract: compatContract, Row: "F1", Action: store.RowActionWrite, Words: "Rate the failure severe.",
		Step:    compatStep,
		Maker:   store.StageMaker{Kind: store.StageMakerOwnerConversation, Quote: "Rate it severe."},
		Session: designSession, At: compatStart + 1,
	}, func(current store.ContractBody) (store.ContractBody, error) {
		return store.ContractBody{
			Body: string(encoded), Decisions: current.Decisions, RowValue: value, SetsRating: true,
		}, nil
	}); err != nil {
		t.Fatalf("WriteContractRow F1: %v", err)
	}
}

// compatFields returns the descriptors of the fields of message named names, and fails the test for a name message
// does not have.
func compatFields(t *testing.T, message proto.Message, names ...protoreflect.Name) []protoreflect.FieldDescriptor {
	t.Helper()
	descriptor := message.ProtoReflect().Descriptor()
	fields := make([]protoreflect.FieldDescriptor, 0, len(names))
	for _, name := range names {
		field := descriptor.Fields().ByName(name)
		if field == nil {
			t.Fatalf("%s has no field %s", descriptor.FullName(), name)
		}
		fields = append(fields, field)
	}
	return fields
}

// requireCompatNumbers fails the test unless each field of message named in numbers has the number it has in the proto
// file. A client reads a field by its number, so a number that moved would read as another field.
func requireCompatNumbers(t *testing.T, message proto.Message, numbers map[protoreflect.Name]protoreflect.FieldNumber) {
	t.Helper()
	for name, number := range numbers {
		if field := compatFields(t, message, name)[0]; field.Number() != number {
			t.Fatalf("%s field %s has number %d, want %d", message.ProtoReflect().Descriptor().FullName(), name,
				field.Number(), number)
		}
	}
}

// compatDecodeWithout decodes message as a client that does not know the fields named in names reads it: the wire bytes
// of those fields are dropped, and the rest are decoded into a fresh message of the same type.
func compatDecodeWithout(t *testing.T, message proto.Message, names ...protoreflect.Name) proto.Message {
	t.Helper()
	fields := compatFields(t, message, names...)
	drop := make([]protowire.Number, 0, len(fields))
	for _, field := range fields {
		drop = append(drop, field.Number())
	}
	raw, err := proto.Marshal(message)
	if err != nil {
		t.Fatalf("Marshal %s: %v", message.ProtoReflect().Descriptor().FullName(), err)
	}
	var kept []byte
	for len(raw) > 0 {
		number, typ, tagLen := protowire.ConsumeTag(raw)
		if tagLen < 0 {
			t.Fatalf("read a tag: %v", protowire.ParseError(tagLen))
		}
		valueLen := protowire.ConsumeFieldValue(number, typ, raw[tagLen:])
		if valueLen < 0 {
			t.Fatalf("read field %d: %v", number, protowire.ParseError(valueLen))
		}
		end := tagLen + valueLen
		if !slices.Contains(drop, number) {
			kept = append(kept, raw[:end]...)
		}
		raw = raw[end:]
	}
	fresh := message.ProtoReflect().New().Interface()
	if err = proto.Unmarshal(kept, fresh); err != nil {
		t.Fatalf("decode %s without its new fields: %v", message.ProtoReflect().Descriptor().FullName(), err)
	}
	return fresh
}

// compatClearedCopy returns a copy of message with the fields named in names cleared.
func compatClearedCopy(t *testing.T, message proto.Message, names ...protoreflect.Name) proto.Message {
	t.Helper()
	copied := proto.Clone(message)
	for _, field := range compatFields(t, message, names...) {
		copied.ProtoReflect().Clear(field)
	}
	return copied
}

// requireCompatMessage fails the test unless got and want are equal messages, and names what they are.
func requireCompatMessage(t *testing.T, where string, got, want proto.Message) {
	t.Helper()
	if !proto.Equal(got, want) {
		t.Fatalf("%s read without its new fields = %v, want %v", where, got, want)
	}
}

// TestServerRestCompatOldClientReadsContractAsBefore reads a contract's Get response and its row write with the new
// fields dropped, as a client that reads none of them does. The response keeps its fields and their numbers, and the
// row write keeps its values and numbers.
func TestServerRestCompatOldClientReadsContractAsBefore(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	compatSeedNewFields(t, st)
	client := contractsClient(t, contractsHandler(t, store.NewReader(path), nil))
	reply, err := client.Get(t.Context(), connect.NewRequest(&orreryv1.ContractsGetRequest{Id: compatContract}))
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	rows := reply.Msg.GetRows()
	if len(rows) != 1 || rows[0].GetStep() != compatStep || len(reply.Msg.GetRated()) != 1 {
		t.Fatalf("new fields rows = %v, rated = %v, want F1's write from step %s and one rated failure",
			rows, reply.Msg.GetRated(), compatStep)
	}

	requireCompatNumbers(t, reply.Msg, map[protoreflect.Name]protoreflect.FieldNumber{
		"contract": 1, "versions": 2, "states": 3, "working": 4, "refusals": 5, "rows": 6, "left": 7, "work": 8,
		"shown": 9, "length": 10,
	})
	requireCompatMessage(t, "ContractsGetResponse", compatDecodeWithout(t, reply.Msg, "rated"),
		compatClearedCopy(t, reply.Msg, "rated"))

	requireCompatNumbers(t, rows[0], map[protoreflect.Name]protoreflect.FieldNumber{
		"seq": 1, "version": 2, "row": 3, "action": 4, "depends": 5, "words": 6, "maker": 7, "time": 8,
	})
	requireCompatMessage(t, "ContractRowWrite", compatDecodeWithout(t, rows[0], "step"), &orreryv1.ContractRowWrite{
		Seq: 1, Version: 1, Row: "F1", Action: store.RowActionWrite, Words: "Rate the failure severe.",
		Maker: &orreryv1.RecordMaker{
			Kind: store.StageMakerOwnerConversation, Quote: "Rate it severe.", Session: designSession,
		},
		Time: compatStart + 1,
	})
}

// TestServerRestCompatOldClientReadsDesignStepAsBefore reads a design step with its became and doing dropped, as a
// client that reads none of them does. The step keeps the values and numbers it had before the epic.
func TestServerRestCompatOldClientReadsDesignStepAsBefore(t *testing.T) {
	t.Parallel()
	st, path := openContractStore(t)
	compatSeedNewFields(t, st)
	got := stepEndsStepOf(t, st, path, compatDesign)
	if len(got.GetBecame()) != 1 || got.GetDoing() != compatDoing {
		t.Fatalf("new fields became = %v, doing = %q, want one row and doing %q", got.GetBecame(), got.GetDoing(),
			compatDoing)
	}

	requireCompatNumbers(t, got, map[protoreflect.Name]protoreflect.FieldNumber{
		"step": 1, "kind": 2, "subject": 3, "status": 4, "report": 5, "verdict": 6, "counted": 7, "created": 8,
		"ended": 9, "reason": 10, "reads": 11, "steelman": 12,
	})
	requireCompatMessage(t, "DesignStep", compatDecodeWithout(t, got, "became", "doing"), &orreryv1.DesignStep{
		Step: compatStep, Kind: store.StepResearch, Subject: "synthetic subject", Status: "running",
		Created: stepEndsStart,
	})
}
