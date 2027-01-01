package protocol_test

import (
	"strings"
	"testing"

	"github.com/joshsymonds/vada/internal/protocol"
)

func TestScopeReviewHints(t *testing.T) {
	t.Parallel()
	for tag, stage := range map[string]string{"cd": "scope", "ce": "arbitration"} {
		id := protocol.NewDeliverySession(stage)
		if !strings.HasPrefix(id, "d311beef"+tag) || protocol.DeliveryRoleHint(id) != stage {
			t.Errorf("%s session %s has hint %q", stage, id, protocol.DeliveryRoleHint(id))
		}
	}
}
