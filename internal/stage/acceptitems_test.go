package stage

import (
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestAcceptOpenItemsAreTheExactStageExceptions(t *testing.T) {
	t.Parallel()
	fx, _ := newStageAcceptFixture(t)
	ctx := t.Context()
	seq := askAcceptQuestion(t, fx, "")
	askAcceptQuestion(t, fx, acceptOther)
	items, err := fx.service.AcceptOpenItems(ctx, acceptContract)
	if err != nil || len(items) != 2 || items[0].Kind != "discovery" || items[0].Ref != "discovery" ||
		!strings.Contains(items[0].Text, "discovery") || items[1].Text != questionText {
		t.Fatalf("missing discovery and shared question: %+v, %v", items, err)
	}
	seedAcceptDiscovery(
		t,
		fx,
		acceptDiscoveryReturn(t, ledgerFinding("S1", acceptContract), ledgerFinding("S2", acceptOther)),
	)
	items, err = fx.service.AcceptOpenItems(ctx, acceptContract)
	want := []store.ContractLeft{
		{Kind: "item", Ref: "S1", Text: "impact of S1"},
		{Kind: "question", Ref: questionName(seq), Text: questionText},
	}
	if err != nil || !slices.Equal(items, want) {
		t.Fatalf("open items = %+v, %v; want %+v", items, err, want)
	}
	if _, err = fx.service.AcceptCheck(ctx, acceptContract, []string{items[0].Ref, items[1].Ref}); err != nil {
		t.Fatalf("listed exceptions do not satisfy acceptance: %v", err)
	}
	answerAcceptQuestion(t, fx, seq)
	disposeAcceptItem(t, fx, "S1", store.DispositionAdopted, "")
	if items, err = fx.service.AcceptOpenItems(ctx, acceptContract); err != nil || len(items) != 0 {
		t.Fatalf("settled items still open: %+v, %v", items, err)
	}
	if _, err = fx.service.AcceptOpenItems(ctx, "missing"); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("unknown agreement: %v", err)
	}
}
