package enginehost

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestParkServedNotNeedingSummaryCarriesTheParkClass shows that the summary of an epic a park holds carries the park's
// class beside its reason. A branch, ref_move or orchestrator park is served as parked, and a release the owner stopped
// keeps its class, so the class each summary names is the one the park was made with.
func TestParkServedNotNeedingSummaryCarriesTheParkClass(t *testing.T) {
	t.Parallel()
	at := time.Unix(1_700_000_000, 0)
	classes := []store.ParkClass{
		store.ParkClassBranch,
		store.ParkClassRefMove,
		store.ParkClassOrchestrator,
		store.ParkClassReleaseOwnerStop,
	}
	for _, class := range classes {
		t.Run(string(class), func(t *testing.T) {
			t.Parallel()
			row := store.ChangeRow{
				ID:         "synthetic-repo/alpha",
				Repository: "synthetic-repo",
				Title:      "synthetic epic",
				Phase:      "accepted",
				Created:    at,
				Changed:    at,
				PhaseAt:    at,
				Parked:     "synthetic park reason",
				ParkClass:  class,
			}
			summary, err := summaryMessage(row)
			if err != nil {
				t.Fatalf("summaryMessage: %v", err)
			}
			if summary.GetParked() != row.Parked {
				t.Errorf("parked = %q, want %q", summary.GetParked(), row.Parked)
			}
			if summary.GetParkClass() != string(class) {
				t.Errorf("park_class = %q, want %q", summary.GetParkClass(), class)
			}
		})
	}
}
