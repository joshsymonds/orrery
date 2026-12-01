package enginehost

import (
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

// reasonedAcceptReason is the reason the conversation gives in the reasoned accept tests, which give no delegation.
const reasonedAcceptReason = "Synthetic reason with no delegation."

// TestAcceptContractReasonedMakerNoDelegation checks that an accept by a conversation maker needs only its reason: an
// accept with a reason and no delegation goes through and stores no delegation, and a blank reason is refused naming
// the reason.
func TestAcceptContractReasonedMakerNoDelegation(t *testing.T) {
	t.Parallel()

	t.Run("goes through with no delegation stored", func(t *testing.T) {
		t.Parallel()
		server := recordsLeftAcceptServer(t)
		proposeUndecided(t, server)
		maker := &v1.StageMaker{Kind: store.StageMakerConversation, Reason: reasonedAcceptReason}
		if err := acceptWithMaker(t.Context(), server.contracts, paneCaller, maker); err != nil {
			t.Fatalf("AcceptContract with a reason and no delegation: %v", err)
		}
		checkRecordsLeftAcceptStates(t, server, &v1.ContractStateChange{
			State: "accepted", Version: 1, By: "session", Session: contractTestPane, Words: contractTestAcceptWords,
			Time:  contractHour(0),
			Maker: &v1.StageMaker{Kind: store.StageMakerConversation, Reason: reasonedAcceptReason},
		})
	})

	t.Run("blank reason refused naming reason", func(t *testing.T) {
		t.Parallel()
		checkContractStateRefusals(t, []contractStateRefusal{{
			name: "conversation with a blank reason and no delegation",
			seed: proposeUndecided,
			call: func(t *testing.T, server contractTestServer) error {
				t.Helper()
				maker := &v1.StageMaker{Kind: store.StageMakerConversation, Reason: "  "}
				return acceptWithMaker(t.Context(), server.contracts, paneCaller, maker)
			},
			code:    connect.CodeInvalidArgument,
			message: "reason: empty",
		}})
	})
}
