package runinfo

import (
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// load returns a pointer to v, for the load fields of an expected Info.
func load(v float64) *float64 { return &v }

// loadText formats a load field for a failure message.
func loadText(p *float64) string {
	if p == nil {
		return "nil"
	}
	return strconv.FormatFloat(*p, 'g', -1, 64)
}

// show formats an Info for a failure message.
func show(info Info) string {
	return fmt.Sprintf("{machine=%q instance=%q load_start=%s load_end=%s}",
		info.Machine, info.Instance, loadText(info.LoadStart), loadText(info.LoadEnd))
}

func TestProcessRunRecordedRunInfo(t *testing.T) {
	t.Run("box file with load_end appended", func(t *testing.T) {
		box := "machine=orrery-gate/64\ninstance=orrery-gate-rdy\nload_start=12.5\n"
		got, err := Parse([]byte(box + "load_end=40\n"))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		want := Info{Machine: "orrery-gate/64", Instance: "orrery-gate-rdy", LoadStart: load(12.5), LoadEnd: load(40)}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Parse = %s, want %s", show(got), show(want))
		}
	})

	t.Run("later line replaces earlier", func(t *testing.T) {
		data := "machine=old\nload_start=1\nmachine=orrery-gate/8\ninstance=a\ninstance=b\nload_start=2.5\n"
		got, err := Parse([]byte(data))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		want := Info{Machine: "orrery-gate/8", Instance: "b", LoadStart: load(2.5)}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Parse = %s, want %s", show(got), show(want))
		}
	})

	t.Run("unknown keys and blank lines ignored", func(t *testing.T) {
		data := "\nhost=gate\n\nmachine=orrery-gate/4\n   \nno equals sign here\nlabel=x\ninstance=i\nload_end=3\n\n"
		got, err := Parse([]byte(data))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		want := Info{Machine: "orrery-gate/4", Instance: "i", LoadEnd: load(3)}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("Parse = %s, want %s", show(got), show(want))
		}
	})

	t.Run("non-numeric load refused", func(t *testing.T) {
		_, err := Parse([]byte("machine=m\nload_start=high\n"))
		if err == nil {
			t.Fatal("Parse of a non-numeric load_start: no error")
		}
		if !strings.Contains(err.Error(), "load_start") {
			t.Fatalf("Parse error %q does not name load_start", err)
		}
	})

	t.Run("empty file", func(t *testing.T) {
		got, err := Parse(nil)
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		if !reflect.DeepEqual(got, Info{}) {
			t.Fatalf("Parse = %s, want empty", show(got))
		}
		if got.Machine != "" || got.Instance != "" || got.LoadStart != nil || got.LoadEnd != nil {
			t.Fatalf("Parse = %s, want empty names and nil loads", show(got))
		}
	})
}
