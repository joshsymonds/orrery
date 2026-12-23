package build

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestIntegrationGroupAfterTasks(t *testing.T) {
	t.Parallel()
	peers := []Peer{
		{Task: store.ChangeTask{Seq: 1, Status: taskOpen, IntegrationGroup: 1}, State: Pending},
		{Task: store.ChangeTask{Seq: 2, Status: taskDone, IntegrationGroup: 1}, State: Pending},
		{Task: store.ChangeTask{Seq: 3, Status: taskOpen, DependsOn: []int64{2}}, State: Pending},
	}
	for _, seq := range []int64{2, 3} {
		if afterRefusal(seq, 1, peers, nil, nil) == "" {
			t.Errorf("allowed T1 to wait for T%d", seq)
		}
	}
	peers[1].State = Integrated
	if afterRefusal(2, 1, peers, nil, nil) != "" {
		t.Error("previously integrated contribution is already available")
	}
}
