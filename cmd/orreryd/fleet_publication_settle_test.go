package main

import "testing"

// awaitControllerSettled waits until the background discovery of out has
// published its snapshot, then returns the newest snapshot. Only a test that
// reads peers, tools or spot services calls it; the constructor itself never
// waits on a peer. It returns when the test's own context ends, so no timer is
// involved.
func awaitControllerSettled(t *testing.T, out ControllerServices) ControllerServices {
	t.Helper()
	select {
	case <-out.Settled():
	case <-t.Context().Done():
		t.Fatal("discovery did not settle before the test ended")
	}
	return out.Current()
}
