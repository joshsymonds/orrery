package grants

import "testing"

// TestRunsElsewhereNamesAnotherMachineThanItsHost checks which reported machines leave no reservation on a run's host: a
// run on a gate box or another host runs elsewhere, and a run that reported its own host, or no machine yet, does not.
func TestRunsElsewhereNamesAnotherMachineThanItsHost(t *testing.T) {
	cases := []struct {
		machine, host string
		want          bool
	}{
		{machine: "orrery-gate/64", host: "vermissian", want: true},
		{machine: "gnomon/16", host: "vermissian", want: true},
		{machine: "vermissian/32", host: "vermissian", want: false},
		{machine: "vermissian", host: "vermissian", want: false},
		{machine: "", host: "vermissian", want: false},
	}
	for _, c := range cases {
		if got := runsElsewhere(c.machine, c.host); got != c.want {
			t.Errorf("runsElsewhere(%q, %q) = %v, want %v", c.machine, c.host, got, c.want)
		}
	}
}
