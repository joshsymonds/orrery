package store

import (
	"context"
	"reflect"
	"testing"
)

// The ids of the design and its two contracts the migration test stores at version 127, before the contract fields.
// The second contract starts after the first.
const (
	contractFieldsDesign = "orrery-0123456/design-compatible"
	contractFieldsFirst  = "orrery-0123456/contract-first"
	contractFieldsSecond = "orrery-0123456/contract-second"
)

// TestContractFieldsCompatibleMigrationReadsOldRows checks 00128_contract_fields.sql on rows stored before it. It opens
// a store at version 127, stores in the old shape a design edge with no reason, an epic's failure with no verb and its
// premise with no survival, and steps the store up to the newest migration. The edge then reads with an empty reason
// beside its after id, the failure with an empty verb and its response unchanged, and the premise with an unset
// survival and its other fields unchanged.
func TestContractFieldsCompatibleMigrationReadsOldRows(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, provider := storeAtVersion(t, 127)
	seedEpic(t, s.db.DB)
	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_failures (epic, position, id, text, rating, response)
		VALUES (?, 0, 'F1', 'The store loses a row', 'serious', 'prevent: R1')`, seededEpic); err != nil {
		t.Fatalf("insert failure: %v", err)
	}
	if _, err := s.fixtureExec(ctx, `INSERT INTO epic_premises (epic, position, id, text, if_wrong)
		VALUES (?, 0, 'P1', 'The store is open', 'Synthetic consequence.')`, seededEpic); err != nil {
		t.Fatalf("insert premise: %v", err)
	}

	titles := map[string]string{
		contractFieldsFirst:  "Contract first",
		contractFieldsSecond: "Contract second",
	}
	for _, contract := range []string{contractFieldsFirst, contractFieldsSecond} {
		if _, err := s.fixtureExec(ctx, `INSERT INTO contracts (id, created) VALUES (?, 1700000300)`,
			contract); err != nil {
			t.Fatalf("insert contract %s: %v", contract, err)
		}
		if _, err := s.fixtureExec(ctx, `INSERT INTO contract_versions
			(contract, version, repository, title, care, body, decisions, open_decisions, words, writer, at,
			changed_rows, changed_sections)
			VALUES (?, 1, '/work/repo', ?, 'serious', '{}', '[]', 0, 'Store the contract',
			'claude-writer', 1700000300, '[]', '[]')`, contract, titles[contract]); err != nil {
			t.Fatalf("insert contract version of %s: %v", contract, err)
		}
		if _, err := s.fixtureExec(ctx, `INSERT INTO contract_states
			(contract, seq, state, version, session, words, at)
			VALUES (?, 1, 'proposed', 1, 'claude-writer', 'Store the contract', 1700000300)`, contract); err != nil {
			t.Fatalf("insert contract state of %s: %v", contract, err)
		}
	}
	if _, err := s.fixtureExec(ctx, `INSERT INTO designs (id, title, conversation, created)
		VALUES (?, 'Design compatible', 'claude-writer', 1700000400)`, contractFieldsDesign); err != nil {
		t.Fatalf("insert design: %v", err)
	}
	if _, err := s.fixtureExec(ctx, `INSERT INTO design_contracts (contract, design, position, added)
		VALUES (?, ?, 1, 1700000400), (?, ?, 2, 1700000400)`,
		contractFieldsFirst, contractFieldsDesign, contractFieldsSecond, contractFieldsDesign); err != nil {
		t.Fatalf("insert design contracts: %v", err)
	}
	// The edge names no reason, as an edge stored before 00128 names none.
	if _, err := s.fixtureExec(ctx, `INSERT INTO design_edges (design, contract, after, created)
		VALUES (?, ?, ?, 1700000400)`, contractFieldsDesign, contractFieldsSecond, contractFieldsFirst); err != nil {
		t.Fatalf("insert design edge: %v", err)
	}

	if _, err := provider.Up(ctx); err != nil {
		t.Fatalf("Up to the newest migration: %v", err)
	}

	design, err := s.Design(ctx, contractFieldsDesign)
	if err != nil {
		t.Fatalf("Design after the Up: %v", err)
	}
	wantContracts := []DesignContract{
		{
			ID: contractFieldsFirst, Title: titles[contractFieldsFirst], Repository: "/work/repo",
			State: ContractProposed, Position: 1,
		},
		{
			ID: contractFieldsSecond, Title: titles[contractFieldsSecond], Repository: "/work/repo",
			State: ContractProposed, Position: 2, After: []string{contractFieldsFirst},
			StartsAfter: []DesignEdgeReason{{After: contractFieldsFirst, Reason: ""}},
		},
	}
	if !reflect.DeepEqual(design.Contracts, wantContracts) {
		t.Fatalf("Design contracts after the Up = %+v, want %+v", design.Contracts, wantContracts)
	}

	epic, err := s.Epic(ctx, seededEpic)
	if err != nil {
		t.Fatalf("Epic after the Up: %v", err)
	}
	wantFailures := []EpicFailure{{
		ID: "F1", Text: "The store loses a row", Rating: "serious", Verb: "", Response: "prevent: R1",
	}}
	if !reflect.DeepEqual(epic.Failures, wantFailures) {
		t.Fatalf("failures after the Up = %+v, want %+v", epic.Failures, wantFailures)
	}
	wantPremises := []EpicPremise{{
		ID: "P1", Text: "The store is open", IfWrong: "Synthetic consequence.", Survives: nil,
	}}
	if !reflect.DeepEqual(epic.Premises, wantPremises) {
		t.Fatalf("premises after the Up = %+v, want %+v", epic.Premises, wantPremises)
	}
}
