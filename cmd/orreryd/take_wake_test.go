package main

import (
	"reflect"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestEpicsOnHostNamesTheEpicsStoredOnTheHost checks that the wake for a host's Take names each epic whose stored host is
// that host, in order, and no other.
func TestEpicsOnHostNamesTheEpicsStoredOnTheHost(t *testing.T) {
	t.Parallel()
	epics := []store.ChangeRow{
		{ID: "repo/one", Host: "vermissian"},
		{ID: "repo/two", Host: ""},
		{ID: "repo/three", Host: "gnomon"},
		{ID: "repo/four", Host: "vermissian"},
	}
	if got, want := epicsOnHost(epics, "vermissian"), []string{"repo/one", "repo/four"}; !reflect.DeepEqual(got, want) {
		t.Errorf("epicsOnHost(vermissian) = %v, want %v", got, want)
	}
	if got := epicsOnHost(epics, "absent"); len(got) != 0 {
		t.Errorf("epicsOnHost(absent) = %v, want none", got)
	}
}
