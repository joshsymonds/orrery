package grants

import (
	"reflect"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// classesStatusClasses returns the classes the status tests give the broker: a fixed class of two hosts, then a launched
// class of the controller that launches its machines.
func classesStatusClasses() []hosts.Class {
	return []hosts.Class{
		{
			Name: "workers", Address: "{name}.example.ts.net:7443", Reach: []string{"ultraviolet"},
			Hosts: []string{"vermissian", "gnomon"},
		},
		{
			Name: "gates", Address: "{name}.example.ts.net:7443", Reach: []string{"gnomon"}, Launcher: "ultraviolet",
			Launch: []string{"launch-gate"}, Retire: []string{"retire-gate"}, List: []string{"list-gates"},
			Limit: 900 * time.Second, Most: 2,
		},
	}
}

// TestClassesStatusCarriesEachClassInFileOrder checks that a broker given the classes the file names reports each of
// them in file order, with no reason, since the file loaded.
func TestClassesStatusCarriesEachClassInFileOrder(t *testing.T) {
	t.Parallel()
	b := NewBroker(Config{})
	t.Cleanup(b.Close)
	want := classesStatusClasses()
	b.SetClasses(want, "")
	status := b.Status()
	if !reflect.DeepEqual(status.Classes, want) {
		t.Fatalf("Status classes = %+v, want %+v", status.Classes, want)
	}
	if status.ClassesErr != "" {
		t.Fatalf("Status classes error = %q, want none for a file that loaded", status.ClassesErr)
	}
}

// TestClassesStatusCarriesReasonWhenFileDoesNotLoad checks that a file which does not load replaces the classes the
// broker held: the status then names no class and gives the reason the file did not load.
func TestClassesStatusCarriesReasonWhenFileDoesNotLoad(t *testing.T) {
	t.Parallel()
	b := NewBroker(Config{})
	t.Cleanup(b.Close)
	b.SetClasses(classesStatusClasses(), "")
	const reason = `classes file /etc/orrery/classes.toml: class "gates": key most: 0 is below 1`
	b.SetClasses(nil, reason)
	status := b.Status()
	if len(status.Classes) != 0 {
		t.Fatalf("Status classes = %+v after a file that did not load, want none", status.Classes)
	}
	if status.ClassesErr != reason {
		t.Fatalf("Status classes error = %q, want %q", status.ClassesErr, reason)
	}
}
