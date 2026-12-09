package stage

import (
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

// TestStepRoleScoutStartsUnderItsRoleName checks that a research step, started through the Stage service, starts under
// the name of the scout role the role file defines, and not under a name of its own.
func TestStepRoleScoutStartsUnderItsRoleName(t *testing.T) {
	t.Parallel()
	fx := newStageResearchFixture(t)
	req := connect.NewRequest(&v1.ResearchRequest{
		Design: stageDesign, Repository: "/repo", Revision: "abc1234", Question: "Does Foo call Bar?",
	})
	req.Header().Set(protocol.HeaderSession, "session-one")
	if _, err := fx.service.Research(t.Context(), req); err != nil {
		t.Fatalf("Research: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one scout start", len(fx.starter.starts))
	}
	if got := fx.starter.starts[0].Agent; got != "scout" {
		t.Fatalf("scout step started under %q, want the scout role's name %q", got, "scout")
	}
}

// TestStepRoleSteelmanStartsUnderItsRoleName checks that a steelman pass, started through the Stage service, starts
// under the name of the steelman role the role file defines.
func TestStepRoleSteelmanStartsUnderItsRoleName(t *testing.T) {
	t.Parallel()
	fx := newStageSteelmanFixture(t)
	proposeSteelmanContract(t, fx, steelmanFixtureContract(steelmanIDA, "Contract A"))
	if _, err := steelmanPass(t, fx, stageDesign, &v1.SteelmanRequest{}); err != nil {
		t.Fatalf("Steelman: %v", err)
	}
	if len(fx.starter.starts) != 1 {
		t.Fatalf("starts = %d, want one steelman start", len(fx.starter.starts))
	}
	if got := fx.starter.starts[0].Agent; got != "steelman" {
		t.Fatalf("steelman step started under %q, want the steelman role's name %q", got, "steelman")
	}
}
