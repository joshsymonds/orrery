package runinfo

import (
	"strings"
	"testing"
)

// TestHeldTimeRunInfoParsesHeldUsec checks that the held_usec key of a run info file is parsed into HeldUsec, and that
// a file without it gives nil. A held_usec value that is not an integer is an error naming the key.
func TestHeldTimeRunInfoParsesHeldUsec(t *testing.T) {
	t.Parallel()
	got, err := Parse([]byte("machine=orrery-gate/64\nheld_usec=750000\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got.HeldUsec == nil || *got.HeldUsec != 750000 {
		t.Fatalf("Parse HeldUsec = %v, want 750000", got.HeldUsec)
	}

	got, err = Parse([]byte("machine=orrery-gate/64\n"))
	if err != nil {
		t.Fatalf("Parse without held_usec: %v", err)
	}
	if got.HeldUsec != nil {
		t.Fatalf("Parse without held_usec HeldUsec = %d, want nil", *got.HeldUsec)
	}

	_, err = Parse([]byte("held_usec=lots\n"))
	if err == nil || !strings.Contains(err.Error(), "held_usec") {
		t.Fatalf("Parse(held_usec=lots) error = %v, want an error naming held_usec", err)
	}
}
