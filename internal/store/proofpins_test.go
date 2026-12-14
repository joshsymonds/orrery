package store

import (
	"context"
	"reflect"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type storedProofSource struct{}

func (storedProofSource) ReadProofBlob(context.Context, string, string, string, string) (string, []byte, bool, error) {
	const data = `version = 1
[[recipes]]
id = "lint"
argv = ["./lint"]
members = [{id="docs",selector="manual"}]
[[obligations]]
id = "manual"
recipe = "lint"
scope = {required=true,phases=["green"]}
witnesses = [{id="links",member="docs",assertion="All links work"}]
`
	return strings.Repeat("c", 40), []byte(data), true, nil
}

func TestProofPinPersistence(t *testing.T) {
	ctx := t.Context()
	st := graphStore(t)
	plan := decideGraph(t, st, graphProposal()).GetPlan()
	rows := executionRows(t, plan.Changes...)
	for i, row := range rows {
		pin, err := proof.Resolve(
			ctx,
			storedProofSource{},
			proof.ResolveRequest{
				Repository: row.Repository,
				Host:       row.Host,
				Base:       row.Base,
				Authority:  "reviewed execution contract " + row.ID,
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		rows[i].ProofPin = pin
	}
	begin := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     plan.Revision,
		Action:   "begin",
		Reason:   "As reviewed",
	}
	start := func() error {
		_, err := st.DecideDelivery(ctx, begin, "owner", "", epicCreated(), rows, emptyDeliveryStage)
		return err
	}
	rows[1].ProofPin.Effective.Obligations[0].Scope.Required = false
	if err := start(); err == nil {
		t.Fatal("stored an unreviewed proof waiver")
	}
	rows[1].ProofPin.Effective.Obligations[0].Scope.Required = true
	rows[1].ProofPin.Base = rows[0].Base
	if err := start(); err == nil {
		t.Fatal("accepted mismatched proof base")
	}
	var count int
	if err := st.read.QueryRowContext(ctx, "SELECT count(*) FROM proof_pins").Scan(&count); err != nil || count != 0 {
		t.Fatal("leaked pin", count, err)
	}
	rows[1].ProofPin.Base = rows[1].Base
	if err := start(); err != nil {
		t.Fatal(err)
	}
	var file string
	if err := st.read.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").
		Scan(&file); err != nil {
		t.Fatal(err)
	}
	restarted, err := Open(ctx, file, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := restarted.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	check := func() {
		t.Helper()
		for _, want := range rows {
			got, readErr := restarted.Epic(ctx, want.ID)
			if readErr != nil || !reflect.DeepEqual(got.ProofPin, want.ProofPin) {
				t.Fatal(got.ProofPin, want.ProofPin, readErr)
			}
		}
	}
	check()
	recut := graphProposal()
	recut.Plan = plan.Revision
	recut.Proposed.Changes[1].After = nil
	decideGraph(t, restarted, recut)
	check()
}
